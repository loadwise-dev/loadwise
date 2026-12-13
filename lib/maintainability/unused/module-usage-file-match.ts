// Bundler calls that load every file matching a literal pattern: Vite's `import.meta.glob(...)` and
// webpack's `require.context(...)`. The matching files are used even though no specifier names them.
import path from 'node:path';
import ts from 'typescript';
import { globExpression } from '../../shared/system/glob.js';
import { isLoaderShadowed, resolvedPath } from './module-usage-dynamic.js';
import type { CallExpression, CompilerOptions, Expression, ObjectLiteralElementLike } from 'typescript';
import type { DynamicLoadSite, ModuleImport, ModuleUsage } from '../types/module-usage.js';
import type { ModuleResolver, SpecifierResolver } from '../types/module-resolver.js';

// Plain data, so a worker thread can send it back. Paths are relative to the scanned project.
export type FileMatch =
  | { kind: 'glob'; include: string[]; exclude: string[] }
  | { kind: 'context'; directory: string; recursive: boolean; source?: string; flags?: string; anyDepth?: boolean };

// A literal call whose files this scan cannot list: everything under `directory` counts as loaded by it.
interface UnmatchedLoad {
  kind: 'unmatched';
  directory: string;
  /** What was written and could not be followed, for the finding's reason. */
  pattern: string;
}

type FileMatchLoad = FileMatch | UnmatchedLoad | 'unresolvable' | undefined;

const relativePattern = /^\.\.?(?:\/|$)/;
// `@/x`, `~/x`, `@@/x`, `~~/x` and `#name/x`: an alias names some project folder this scan cannot resolve, but what
// follows it must still end the path of every file it loads.
const aliasHead = /^(?:@@?|~~?|#[\w.-]+)\/(.*)$/;
// The pattern and the file names it runs against both come from the scanned repository. A pattern inside
// this budget has no nested groups, backreferences or lookarounds, a bounded number of groups,
// alternatives and variable terms, and meets only paths up to MAX_MATCHED_PATH_LENGTH; anything else is
// not run.
const MAX_PATTERN_LENGTH = 200;
const MAX_GROUPS = 3;
// Each alternative inside a group is one more branch the engine retries on failure.
const MAX_GROUP_ALTERNATIONS = 8;
// A quantifier whose repeat count can vary by more than one multiplies the backtracking: adjacent `.{0,30}` terms
// cost n^k. Optional `?` terms double it each. A fixed `{n}` repeat adds no choices.
const MAX_VARIABLE_QUANTIFIERS = 2;
// An unanchored pattern is retried from every start position of the path, so each variable term costs one
// more power of the path length on top of that.
const MAX_UNANCHORED_VARIABLE_QUANTIFIERS = 1;
const MAX_OPTIONAL_QUANTIFIERS = 3;
// A longer path is not run against the pattern and counts as matched, the conservative answer.
const MAX_MATCHED_PATH_LENGTH = 128;
// The parts of a pattern the budget cares about; escapes and character classes are matched so that what
// they contain is not mistaken for a group or a quantifier. A group's own `?:` or `?<name>` is part of its
// opening, and a `?` after a quantifier is the lazy modifier.
const budgetToken =
  /(?<backReference>\\(?:[1-9]|k<))|\\.|(?<classStart>\[)|(?<classEnd>\])|(?<lookaround>\(\?(?:=|!|<=|<!))|(?<open>\((?:\?(?::|<))?)|(?<close>\)[*+?{]?)|(?<alternation>\|)|(?<quantifier>[*+]|\{\d+(?:,\d*)?\}|\?)\??/gs;
const ignoredRegexFlags = /[gy]/g;

function isImportMetaGlob(callee: Expression): boolean {
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'glob' &&
    ts.isMetaProperty(callee.expression) &&
    callee.expression.keywordToken === ts.SyntaxKind.ImportKeyword
  );
}

function isRequireContext(callee: Expression): boolean {
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'context' &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'require' &&
    !isLoaderShadowed(callee.expression)
  );
}

function literalStrings(argument: Expression): string[] | undefined {
  const target = resolvedPath(ts.skipOuterExpressions(argument));
  if (ts.isStringLiteralLike(target)) return [target.text];
  if (!ts.isArrayLiteralExpression(target)) return;
  const elements = target.elements.map((element) => ts.skipOuterExpressions(element));
  if (elements.every(ts.isStringLiteralLike)) return elements.map((element) => element.text);
}

// Vite's `base` option moves what patterns are relative to, and a spread or computed key can hide it.
function mayChangeGlobBase(property: ObjectLiteralElementLike): boolean {
  if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return true;
  if (!ts.isIdentifier(property.name) && !ts.isStringLiteral(property.name)) return true;
  return property.name.text === 'base';
}

function unmatchedLoad(directory: string, pattern: string): UnmatchedLoad {
  return { kind: 'unmatched', directory, pattern };
}

/**
 * The project-relative paths a tsconfig `paths` alias maps a specifier or glob pattern to, or undefined when no
 * alias applies or a target leaves the scanned project.
 */
export type AliasPaths = (specifier: string) => string[] | undefined;

interface PathsMatch {
  prefix: string;
  captured: string;
  targets: string[];
}

// TypeScript's rule: of the `paths` keys whose `prefix*suffix` shape fits, the longest prefix wins. A bare `*`
// key is skipped: it would claim every alias a bundler defines on its own.
function longestPathsMatch(specifier: string, paths: NonNullable<CompilerOptions['paths']>): PathsMatch | undefined {
  if (Object.hasOwn(paths, specifier) && !specifier.includes('*'))
    return { prefix: specifier, captured: '', targets: paths[specifier] };
  let best: PathsMatch | undefined;
  for (const [key, targets] of Object.entries(paths)) {
    const [prefix, suffix, ...rest] = key.split('*');
    if (!prefix || suffix === undefined || rest.length) continue;
    const fits = specifier.length >= key.length - 1 && specifier.startsWith(prefix) && specifier.endsWith(suffix);
    if (!fits || (best && best.prefix.length >= prefix.length)) continue;
    best = { prefix, captured: specifier.slice(prefix.length, specifier.length - suffix.length), targets };
  }
  return best;
}

/**
 * Follows specifiers through the `paths` aliases of the file's tsconfig, such as `@modules/*.ts` to
 * `src/modules/*.ts` for `"@modules/*": ["./src/modules/*"]`. Only a resolver that knows compiler options can.
 */
export function tsconfigAliasPaths(
  resolve: SpecifierResolver & Partial<Pick<ModuleResolver, 'optionsFor'>>,
  fileAbsolute: string,
  file: string,
): AliasPaths | undefined {
  const options = resolve.optionsFor?.(fileAbsolute);
  const paths = options?.paths;
  const base = options?.baseUrl ?? options?.pathsBasePath;
  if (!paths || typeof base !== 'string') return;
  // `file` is the project-relative form of `fileAbsolute`, so stepping up once per segment reaches the root.
  const root = path.resolve(fileAbsolute, ...file.split('/').map(() => '..'));
  return (specifier) => {
    const match = longestPathsMatch(specifier, paths);
    if (!match || match.targets.some((target) => target.split('*').length > 2)) return;
    const mapped = match.targets.map((target) =>
      path
        .relative(
          root,
          path.resolve(
            base,
            target.replaceAll('*', () => match.captured),
          ),
        )
        .replaceAll(path.sep, '/'),
    );
    if (mapped.every((target) => target !== '..' && !target.startsWith('../') && !path.isAbsolute(target)))
      return mapped;
  };
}

// `./a/*.ts` beside the file, or `/a/*.ts` from the root of the package that holds it, which stays
// root-absolute here until the matcher knows the package. An alias pattern matches its tail at any depth,
// unless nothing but wildcards follows the alias. A bare pattern could point anywhere.
function patternGlobs(
  pattern: string,
  file: string,
  aliasPaths: AliasPaths | undefined,
  negated: boolean,
): string[] | undefined {
  if (pattern.startsWith('/')) return [path.posix.normalize(pattern)];
  if (relativePattern.test(pattern)) return [path.posix.join(path.posix.dirname(file), pattern)];
  const mapped = aliasPaths?.(pattern);
  if (mapped) return mapped;
  // A widened exclusion could erase evidence of files a positive pattern actually loads.
  if (negated) return [];
  const aliasTail = aliasHead.exec(pattern)?.[1];
  if (aliasTail !== undefined && /[^*/]/.test(aliasTail)) return ['**/' + aliasTail];
}

function globLoad(call: CallExpression, file: string, aliasPaths: AliasPaths | undefined): FileMatchLoad {
  const [patterns, options] = call.arguments.map((argument) => ts.skipOuterExpressions(argument));
  const written = patterns && literalStrings(patterns);
  if (!written) return 'unresolvable';
  const description = written.join(', ');
  if (options && (!ts.isObjectLiteralExpression(options) || options.properties.some(mayChangeGlobBase)))
    return unmatchedLoad('.', description);
  const include: string[] = [];
  const exclude: string[] = [];
  for (const pattern of written) {
    const negated = pattern.startsWith('!');
    const resolved = patternGlobs(negated ? pattern.slice(1) : pattern, file, aliasPaths, negated);
    if (resolved === undefined) return unmatchedLoad('.', description);
    (negated ? exclude : include).push(...resolved);
  }
  return include.length ? { kind: 'glob', include, exclude } : 'unresolvable';
}

type QuantifierKind = 'variable' | 'optional' | 'fixed';

function quantifierKind(quantifier: string): QuantifierKind {
  if (quantifier === '?') return 'optional';
  const range = /^\{(\d+)(?:(,)(\d*))?\}$/.exec(quantifier);
  if (!range) return 'variable';
  const [, minimum = '', comma, maximum] = range;
  if (!comma) return 'fixed';
  if (maximum === '') return 'variable';
  if (maximum === minimum) return 'fixed';
  return minimum === '0' && maximum === '1' ? 'optional' : 'variable';
}

// Track delimiters in one pass so unmatched opening brackets never rescan the rest of the pattern.
function* budgetTokens(source: string) {
  let insideClass = false;
  for (const { groups: token = {} } of source.matchAll(budgetToken)) {
    if (insideClass) {
      if (token.classEnd) insideClass = false;
    } else if (token.classStart) insideClass = true;
    else yield token;
  }
}

function isWithinBacktrackingBudget(source: string): boolean {
  if (source.length > MAX_PATTERN_LENGTH) return false;
  let groups = 0;
  let variable = 0;
  let optional = 0;
  let alternations = 0;
  let insideGroup = false;
  // A top-level `|` leaves the leading `^` covering only the first branch.
  let anchored = source.startsWith('^');
  for (const token of budgetTokens(source)) {
    if (token.backReference || token.lookaround) return false;
    if (token.alternation && !insideGroup) anchored = false;
    if (token.alternation && insideGroup && ++alternations > MAX_GROUP_ALTERNATIONS) return false;
    if (token.open) {
      if (insideGroup || ++groups > MAX_GROUPS) return false;
      insideGroup = true;
    }
    if (token.close) {
      if (token.close.length > 1) return false;
      insideGroup = false;
    }
    if (!token.quantifier) continue;
    const kind = quantifierKind(token.quantifier);
    if (kind === 'variable' && ++variable > MAX_VARIABLE_QUANTIFIERS) return false;
    if (kind === 'optional' && ++optional > MAX_OPTIONAL_QUANTIFIERS) return false;
  }
  return anchored || variable <= MAX_UNANCHORED_VARIABLE_QUANTIFIERS;
}

function isSafeRegex(source: string, flags: string): boolean {
  if (!isWithinBacktrackingBudget(source)) return false;
  try {
    new RegExp(source, flags);
    return true;
  } catch {
    return false;
  }
}

// `./` and `./sub/` are webpack's documented forms; a trailing slash would double up in the match prefix.
function contextDirectory(file: string, written: string): string {
  return path.posix.join(path.posix.dirname(file), written).replace(/(?<=.)\/$/, '');
}

// `require.context(directory, useSubdirectories = true, regExp = /^\.\/.*$/)`.
function contextLoad(call: CallExpression, file: string): FileMatchLoad {
  const [directory, recursive, expression] = call.arguments.map((argument) => ts.skipOuterExpressions(argument));
  if (!directory || !ts.isStringLiteralLike(directory)) return 'unresolvable';
  const anyDepth = !relativePattern.test(directory.text);
  const aliasTail = anyDepth ? aliasHead.exec(directory.text)?.[1]?.replace(/\/$/, '') : undefined;
  // A bare directory, or an alias with nothing after it, could be anywhere in the project.
  if (anyDepth && !aliasTail) return unmatchedLoad('.', directory.text);
  const scope = aliasTail ?? contextDirectory(file, directory.text);
  // An alias folder cannot be named as one scope, so what the call cannot be followed on widens the match
  // to every file of those folders instead.
  const unfollowed = (pattern: string, match: FileMatch) => (anyDepth ? match : unmatchedLoad(scope, pattern));
  const match: FileMatch = {
    kind: 'context',
    directory: scope,
    recursive: recursive?.kind !== ts.SyntaxKind.FalseKeyword,
    ...(anyDepth && { anyDepth }),
  };
  if (recursive && recursive.kind !== ts.SyntaxKind.TrueKeyword && recursive.kind !== ts.SyntaxKind.FalseKeyword)
    return unfollowed(directory.text, { ...match, recursive: true });
  if (!expression) return match;
  if (!ts.isRegularExpressionLiteral(expression)) return unfollowed(directory.text, match);
  const split = expression.text.lastIndexOf('/');
  const source = expression.text.slice(1, split);
  const flags = expression.text.slice(split + 1).replaceAll(ignoredRegexFlags, '');
  return isSafeRegex(source, flags) ? { ...match, source, flags } : unfollowed(expression.text, match);
}

/**
 * What a bundler pattern call loads, `'unresolvable'` when its argument is not a literal this scan can
 * follow, or undefined for any other call.
 */
export function fileMatchLoad(call: CallExpression, file: string, aliasPaths?: AliasPaths): FileMatchLoad {
  const callee = call.expression;
  if (isImportMetaGlob(callee)) return globLoad(call, file, aliasPaths);
  if (isRequireContext(callee)) return contextLoad(call, file);
}

// Sits in the folder of the file that calls it, so it never counts as a load from anywhere.
export function fileMatchSite(
  position: { line: number; column: number },
  file: string,
  fileMatch: FileMatch,
): DynamicLoadSite {
  return { ...position, directory: path.posix.dirname(file), fileMatch };
}

/** The site a pattern call leaves: its matcher, or the folder whose files it may load. */
export function patternCallSite(
  position: { line: number; column: number },
  file: string,
  load: FileMatch | UnmatchedLoad | 'unresolvable',
): DynamicLoadSite {
  if (load === 'unresolvable') return position;
  if (load.kind !== 'unmatched') return fileMatchSite(position, file, load);
  return { ...position, directory: load.directory, unresolvedPattern: load.pattern };
}

// The nearest package folder above the file, which a root-absolute glob is resolved against.
function packageDirectoryOf(file: string, packageDirectories: readonly string[]): string {
  let nearest = '';
  for (const directory of packageDirectories)
    if (file.startsWith(directory + '/') && directory.length > nearest.length) nearest = directory;
  return nearest;
}

function createMatcher(match: FileMatch, packageDirectory: string): (candidate: string) => boolean {
  if (match.kind === 'glob') {
    const inPackage = (pattern: string) =>
      globExpression(pattern.startsWith('/') ? path.posix.join(packageDirectory, pattern.slice(1)) : pattern, {
        characterClasses: true,
      });
    const include = match.include.map(inPackage);
    const exclude = match.exclude.map(inPackage);
    return (candidate) =>
      include.some((pattern) => pattern.test(candidate)) && !exclude.some((pattern) => pattern.test(candidate));
  }
  const prefix = match.directory === '.' ? '' : match.directory + '/';
  const expression = match.source === undefined ? undefined : new RegExp(match.source, match.flags);
  const { recursive } = match;
  function matchesInside(inside: string): boolean {
    if (!recursive && inside.includes('/')) return false;
    if (inside.length > MAX_MATCHED_PATH_LENGTH) return true;
    return expression === undefined || expression.test('./' + inside);
  }
  if (match.anyDepth) {
    const marker = '/' + prefix;
    return (candidate) => {
      const padded = '/' + candidate;
      for (let at = padded.indexOf(marker); at !== -1; at = padded.indexOf(marker, at + 1))
        if (matchesInside(candidate.slice(at + prefix.length))) return true;
      return false;
    };
  }
  return (candidate) => candidate.startsWith(prefix) && matchesInside(candidate.slice(prefix.length));
}

interface DistinctPattern {
  fileMatch: FileMatch;
  packageDirectory: string;
  callers: Set<string>;
}

// Identical pattern calls load the same files, so a generated project repeating one call thousands of times
// still matches it once.
function distinctPatterns(
  files: readonly string[],
  usages: readonly ModuleUsage[],
  packageDirectories: readonly string[],
): Iterable<DistinctPattern> {
  const patterns = new Map<string, DistinctPattern>();
  usages.forEach(({ dynamicUnresolved }, position) => {
    for (const { fileMatch } of dynamicUnresolved) {
      if (!fileMatch) continue;
      const packageDirectory = packageDirectoryOf(files[position], packageDirectories);
      const key = JSON.stringify([packageDirectory, fileMatch]);
      const pattern = patterns.get(key) ?? { fileMatch, packageDirectory, callers: new Set<string>() };
      pattern.callers.add(files[position]);
      patterns.set(key, pattern);
    }
  });
  return patterns.values();
}

/** Every project file the scanned files' pattern calls load, as imports of all their exports. */
export function fileMatchImports(
  files: readonly string[],
  usages: readonly ModuleUsage[],
  packageDirectories: readonly string[] = [],
): ModuleImport[] {
  const imports: ModuleImport[] = [];
  let remaining: Set<string> | undefined;
  for (const { fileMatch, packageDirectory, callers } of distinctPatterns(files, usages, packageDirectories)) {
    const matches = createMatcher(fileMatch, packageDirectory);
    // A call does not load the file it is written in, but the same pattern called elsewhere does.
    const loadsFile = (candidate: string) => callers.size > 1 || !callers.has(candidate);
    // Every match imports all exports. Later patterns can only add previously unmatched files.
    remaining ??= new Set(files);
    for (const candidate of remaining) {
      if (!loadsFile(candidate) || !matches(candidate)) continue;
      imports.push({ to: candidate, names: 'all' });
      remaining.delete(candidate);
    }
    if (!remaining.size) break;
  }
  return imports;
}
