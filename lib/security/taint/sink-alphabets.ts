// Which allowlist patterns close a value for a sink. The general closed-alphabet check
// (pg-identifier-guards) rejects a dot or a space because some sinks give them meaning, but accepts
// `*`, `(` and `)`. For the sinks below a pattern closes the value only when it can match none of the
// characters that sink treats as syntax, and a single character class such as `/^[a-zA-Z0-9_.%]+$/`
// qualifies even when the general check rejects it.
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { isClosedAnchoredRegex, isValidation } from '../pg-identifier-guards.js';
import { onlyRegexCalls } from './filename-guard.js';
import type { Expression, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, SinkKind } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

// Shell metacharacters, quotes, globs, whitespace (argument splitting) and cmd.exe's `^`.
const shellSyntax = ' \t\r\n\v\f;&|`$()<>\\\'"*?[]{}~!#^';
// RFC 4515 filter syntax.
const ldapFilterSyntax = '*()\\\0';
// Calls and template literals in evaluated code.
const codeSyntax = '()`';
// A value stored in application-wide state has no syntax: any readable anchored allowlist bounds it.
// Path separators, drive colon and NUL: without them a value stays one path segment, so it cannot
// leave the directory it is appended to (a lone `..` names a directory, not a file).
const pathSyntax = '/\\:\0';
// Whitespace, quotes, brackets, parentheses, operators, union, attribute and variable markers start
// new expression or operator syntax.
const xpathSyntax = ' \t\r\n\v\f\'"[]()/@=|<>$,*!:';
const sinkSyntax: Partial<Record<SinkKind, string>> = {
  shell: shellSyntax,
  ldap: ldapFilterSyntax,
  code: codeSyntax,
  'trust-boundary': '',
  path: pathSyntax,
  xpath: xpathSyntax,
};
// Sinks whose listed syntax is complete, so a single class that leaves it out closes the value even
// with a dot or a space. Evaluated code has more syntax than its list (property access, operators).
const singleClassSinks = new Set<SinkKind>(['shell', 'ldap', 'trust-boundary', 'path', 'xpath']);

// `^[class]+$`, `^[class]*$` or `^[class]{n,m}$`, with no flag other than `i`.
const singleClassPattern = /^\/\^\[([^\]^][^\]]*)\](?:[+*]|\{\d+(?:,\d*)?\})\$\/i?$/;
const quantifierBraces = /^\{\d+(?:,\d*)?\}/;
const patternSyntax = '^$()|?*+';
const escapedLiteral = /[\\^$.*+?()[\]{}|/-]/;
const classEscapes: Record<string, string> = {
  d: '0123456789',
  w: 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_',
  s: ' \t\r\n\v\f',
};

// The characters of one class item and the index after it, or undefined for an escape it cannot
// bound (`\S`, `\x41`, `\p{L}`, `\b`).
function classItem(body: string, index: number): [string, number] | undefined {
  if (body[index] !== '\\') return [body[index], index + 1];
  const escaped = body[index + 1];
  if (escaped === undefined) return;
  if (classEscapes[escaped]) return [classEscapes[escaped], index + 2];
  return escapedLiteral.test(escaped) ? [escaped, index + 2] : undefined;
}

// Whether the class can match any of `forbidden`; undefined when the class cannot be read.
function classAllows(body: string, forbidden: string): boolean | undefined {
  for (let index = 0; index < body.length;) {
    const item = classItem(body, index);
    if (!item) return;
    const [start, next] = item;
    if (body[next] === '-' && next + 1 < body.length && start.length === 1) {
      const end = classItem(body, next + 1);
      if (!end || end[0].length !== 1) return;
      const [low, high] = [start.codePointAt(0) ?? 0, end[0].codePointAt(0) ?? 0];
      if ([...forbidden].some((char) => (char.codePointAt(0) ?? -1) >= low && (char.codePointAt(0) ?? -1) <= high))
        return true;
      index = end[1];
      continue;
    }
    if ([...start].some((char) => forbidden.includes(char))) return true;
    index = next;
  }
  return false;
}

// The index of the `]` closing the class opened at `start`, skipping escapes.
function classEnd(source: string, start: number) {
  for (let index = start + 1; index < source.length; index++) {
    if (source[index] === '\\') index++;
    else if (source[index] === ']') return index;
  }
  return -1;
}

// The index after the `)` closing the group opened at `start`, skipping escapes and classes.
function groupEnd(source: string, start: number) {
  let depth = 0;
  let index = start;
  while (index < source.length) {
    if (source[index] === '\\') index++;
    else if (source[index] === '[') index = classEnd(source, index);
    else if (source[index] === '(') depth++;
    else if (source[index] === ')' && --depth === 0) return index + 1;
    if (index < 0) return -1;
    index++;
  }
  return -1;
}

// The index after the `(?` group opening at `start`, or undefined for a group that cannot be read.
// A lookahead such as `(?!root$)` consumes nothing, so the characters it names never reach the value
// and the whole group is skipped. A non-capturing or named group is read from its body on;
// lookbehinds are not read.
function specialGroupNext(source: string, start: number): number | undefined {
  const kind = source[start + 2];
  if (kind === ':') return start + 3;
  const name = kind === '<' ? /^\(\?<[A-Za-z_$][\w$]*>/.exec(source.slice(start)) : undefined;
  if (name) return start + name[0].length;
  if (kind !== '=' && kind !== '!') return;
  const end = groupEnd(source, start);
  return end < 0 ? undefined : end;
}

// Whether a pattern source can match any of `forbidden`; undefined when it cannot be read.
function sourceAllows(source: string, forbidden: string): boolean | undefined {
  for (let index = 0; index < source.length;) {
    const char = source[index];
    if (char === '[') {
      const end = classEnd(source, index);
      const body = source.slice(index + 1, end);
      if (end < 0 || body.startsWith('^')) return;
      const allows = classAllows(body, forbidden);
      if (allows !== false) return allows;
      index = end + 1;
    } else if (char === '\\') {
      const item = classItem(source, index);
      if (!item) return;
      if ([...item[0]].some((literal) => forbidden.includes(literal))) return true;
      index = item[1];
    } else if (char === '(' && source[index + 1] === '?') {
      const next = specialGroupNext(source, index);
      if (next === undefined) return;
      index = next;
    } else if (char === '{' && quantifierBraces.test(source.slice(index))) {
      index = source.indexOf('}', index) + 1;
    } else if (patternSyntax.includes(char)) {
      index++;
    } else {
      if (forbidden.includes(char)) return true;
      index++;
    }
  }
  return false;
}

function immutableRegexLiteral(node: Expression, checker: CheckerAdapter): Expression | undefined {
  let pattern = unwrapExpression(node);
  if (!ts.isIdentifier(pattern)) return ts.isRegularExpressionLiteral(pattern) ? pattern : undefined;
  const declaration: VariableDeclaration | undefined = checker
    .getSymbolAtLocation(pattern)
    ?.declarations?.find(ts.isVariableDeclaration);
  if (!declaration || !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) || !onlyRegexCalls(declaration)) return;
  pattern = constInitializer(pattern, checker) ?? pattern;
  return ts.isRegularExpressionLiteral(pattern) ? pattern : undefined;
}

/**
 * Whether an allowlist pattern closes the value for `sinkKind`: a closed anchored pattern, and for a
 * sink with listed syntax, one that can match none of that syntax (for shell, LDAP and trust-boundary
 * sinks, also a single class the closed check rejects).
 */
function closesForSink(node: Expression, sinkKind: SinkKind | undefined, checker: CheckerAdapter): boolean {
  // A format check does not make comparing an authentication secret constant time.
  if (sinkKind === 'secret-comparison') return false;
  const forbidden = sinkKind && sinkSyntax[sinkKind];
  if (!sinkKind || forbidden === undefined) return isClosedAnchoredRegex(node, checker);
  const pattern = immutableRegexLiteral(node, checker);
  if (!pattern || !ts.isRegularExpressionLiteral(pattern)) return false;
  const literal = pattern.text;
  const readable =
    isClosedAnchoredRegex(pattern, checker) || (singleClassSinks.has(sinkKind) && singleClassPattern.test(literal));
  if (!readable || sourceAllows(literal.slice(1, literal.lastIndexOf('/')), forbidden) !== false) return false;
  return sinkKind !== 'path' || matchesNoDotSegment(literal);
}

// A lone `.` or `..` is a path segment that climbs or stays, so `path.join(base, '..')` escapes one
// level. A pattern that cannot be built, or that matches either, does not close the value.
function matchesNoDotSegment(literal: string): boolean {
  const flagStart = literal.lastIndexOf('/');
  try {
    const pattern = new RegExp(literal.slice(1, flagStart), literal.slice(flagStart + 1).replaceAll(/[gy]/g, ''));
    return !pattern.test('.') && !pattern.test('..');
  } catch {
    return false;
  }
}

// Whether a schema `pattern(regex, options)` call keeps the allowlist meaning: no options, a name or
// message, or an options object without `invert` (Joi's `{ invert: true }` means "must not match").
// A `const` is judged by its initializer.
function keepsMatchMeaning(options: Expression | undefined, checker: CheckerAdapter): boolean {
  let value = options && unwrapExpression(options);
  if (value && ts.isIdentifier(value)) value = constInitializer(value, checker) ?? value;
  if (!value || ts.isStringLiteralLike(value) || ts.isTemplateExpression(value)) return true;
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return true;
  if (!ts.isObjectLiteralExpression(value)) return false;
  return value.properties.every((property) => {
    const key = property.name;
    // A spread or computed key can hide `invert`.
    if (!key || !(ts.isIdentifier(key) || ts.isStringLiteral(key))) return false;
    if (key.text !== 'invert') return true;
    return ts.isPropertyAssignment(property) && property.initializer.kind === ts.SyntaxKind.FalseKeyword;
  });
}

// `pattern.test(name)` with a pattern that closes the value for `sinkKind`, or a literal-list check.
function sinkValidation(condition: Expression, name: string, sinkKind: SinkKind | undefined, checker: CheckerAdapter) {
  const call = unwrapExpression(condition);
  const callee = ts.isCallExpression(call) ? unwrapExpression(call.expression) : undefined;
  if (!callee || !ts.isPropertyAccessExpression(callee) || callee.name.text !== 'test')
    return isValidation(condition, name, checker);
  return (
    ts.isCallExpression(call) && call.arguments.length === 1 && closesForSink(callee.expression, sinkKind, checker)
  );
}

export { closesForSink, keepsMatchMeaning, sinkValidation };
