// Values that cannot carry injectable text (design section 2.4).
import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { isBuiltinReference, isGuardedUse } from './guards.js';
import type { CallExpression, Expression, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SinkKind, TypeAdapter } from '../../shared/types.js';

// Functions whose result is a number or boolean for every input.
const numericFunctions = new Set(['Number', 'parseInt', 'parseFloat', 'BigInt', 'Boolean']);
const rfc4515RequiredEscapes = ['\\', '*', '(', ')'];

// A name that a project declaration shadows (`const parseInt = (v) => v`) is not the built-in and
// earns no credit.
function isNumericCall(call: CallExpression, checker: CheckerAdapter) {
  return isNumericFunction(call.expression, checker);
}

// `Number`, `parseInt`, `Math.round` and the other built-ins `isNumericCall` accepts, called or
// passed as a callback.
function isNumericFunction(expression: Expression, checker: CheckerAdapter) {
  const callee = ts.skipOuterExpressions(expression);
  const isBuiltin = (identifier: Identifier) => isBuiltinReference(identifier, checker);
  if (ts.isIdentifier(callee)) return numericFunctions.has(callee.text) && isBuiltin(callee);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    (callee.expression.text === 'Math' ||
      (callee.expression.text === 'Number' && ['parseInt', 'parseFloat'].includes(callee.name.text))) &&
    isBuiltin(callee.expression)
  );
}

function isDate(type: TypeAdapter) {
  return type.getSymbol()?.name === 'Date';
}

function scalarOnly(type: TypeAdapter): boolean {
  const flags = ts.TypeFlags;
  if (type.isUnion()) return (type.types ?? []).every(scalarOnly);
  if (
    type.flags &
    (flags.NumberLike | flags.BigIntLike | flags.BooleanLike | flags.EnumLike | flags.Null | flags.Undefined)
  )
    return true;
  return !!(type.flags & flags.StringLiteral) || isDate(type);
}

// A resolved number, bigint, boolean, enum, Date or string-literal union. any, unknown and
// unresolved types never prune, so missing packages can only remove pruning, never add it.
function isPrunedType(node: Node, checker: CheckerAdapter) {
  const type = checker.getTypeAtLocation(node);
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Never)) return false;
  if (
    type.isUnion() &&
    (type.types ?? []).every((member) => member.flags & (ts.TypeFlags.Null | ts.TypeFlags.Undefined))
  )
    return false;
  return scalarOnly(type);
}

// The subject passed a guard that pins its value before `use` (see guards.ts), and is not
// reassigned.
function isGuarded(subject: Expression, use: Node, checker: CheckerAdapter, sinkKind?: SinkKind) {
  return isGuardedUse(subject, use, checker, sinkKind === 'path', sinkKind);
}

// Sink kinds where a string can do no harm, only an object (`{ "$ne": null }`).
function stringIsSafe(sinkKind: SinkKind) {
  return sinkKind === 'nosql';
}

function couldBeString(node: Node, checker: CheckerAdapter) {
  const type = checker.getTypeAtLocation(node);
  const stringFlags = ts.TypeFlags.StringLike | ts.TypeFlags.Any | ts.TypeFlags.Unknown;
  return (type.isUnion() ? (type.types ?? []) : [type]).some((member) => member.flags & stringFlags);
}

const REQUIRED_REGEX_METACHARS = [...'.*+?^${}()|[]\\'];

function hasAllRegexMetacharacters(literalText: string): boolean {
  const lastSlash = literalText.lastIndexOf('/');
  if (lastSlash <= 1) return false;
  const body = literalText.slice(1, lastSlash);
  const flags = literalText.slice(lastSlash + 1);
  if (!flags.includes('g') || flags.includes('y') || !body.startsWith('[') || !body.endsWith(']')) return false;
  const inner = body.slice(1, -1);
  if (!inner || inner.startsWith('^')) return false;
  const covered = new Set<string>();
  for (let i = 0; i < inner.length;) {
    const ch = inner[i];
    if (ch === '\\') {
      if (i + 1 >= inner.length) return false;
      covered.add(inner[i + 1]);
      i += 2;
      continue;
    }
    if (ch === ']') return false;
    if (ch === '-' && i > 0 && i + 1 < inner.length) return false;
    covered.add(ch);
    i += 1;
  }
  return REQUIRED_REGEX_METACHARS.every((meta) => covered.has(meta));
}

// Recognize `RegExp.escape(...)` and full metacharacter `.replace()` / `.replaceAll()` escapes
// without evaluating a regex from source under review.
function isRegexEscape(call: CallExpression, checker: CheckerAdapter) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  if (
    callee.name.text === 'escape' &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'RegExp' &&
    call.arguments.length >= 1 &&
    isBuiltinReference(callee.expression, checker)
  ) {
    return true;
  }
  if (callee.name.text !== 'replace' && callee.name.text !== 'replaceAll') return false;
  const [pattern, replacement] = call.arguments;
  return (
    pattern &&
    ts.isRegularExpressionLiteral(pattern) &&
    hasAllRegexMetacharacters(pattern.text) &&
    replacement &&
    ts.isStringLiteralLike(replacement) &&
    replacement.text === '\\$&' &&
    couldBeString(callee.expression, checker)
  );
}

// Recognize RFC 4515 LDAP filter escaping: global .replace() covering \, *, (, ), and NUL (\0/\x00/\u0000),
// or ldap-escape's `filter` helper (distinct from `dn` escaping).
function isRfc4515CharClass(patternText: string): boolean {
  const match = patternText.match(/^\/\[((?:\\.|[^\]\\])+)\]\/([dgimsuv]*)$/);
  if (!match || !match[2].includes('g')) return false;
  const body = match[1];
  if (match[2].includes('v') && (body.includes('&&') || body.includes('--'))) return false;
  if (body.startsWith('^')) return false;
  const unescaped = body.replaceAll('\\\\', '\u0001');
  const hasNul = /\\(?:0(?!\d)|x00|u0000)/.test(unescaped) || (/[uv]/.test(match[2]) && /\\u\{0+\}/.test(unescaped));
  if (!hasNul) return false;
  return rfc4515RequiredEscapes.every((ch) => (ch === '\\' ? body.includes('\\\\') : unescaped.includes(ch)));
}

function isLdapEscapeModuleMember(expression: Expression, member: 'filter' | 'dn', checker: CheckerAdapter): boolean {
  const node = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(node)) {
    const binding = importedFrom(node, checker);
    return binding?.module === 'ldap-escape' && binding.exported === member;
  }
  if (ts.isPropertyAccessExpression(node) && node.name.text === member && ts.isIdentifier(node.expression)) {
    const binding = importedFrom(node.expression, checker);
    return binding?.module === 'ldap-escape' && (binding.exported === '*' || binding.exported === 'default');
  }
  return false;
}

function isLdapFilterTag(tag: Expression, checker: CheckerAdapter): boolean {
  return isLdapEscapeModuleMember(tag, 'filter', checker);
}

function methodReceiver(node: Expression, method: string, expected: readonly (string | number)[]) {
  if (
    !ts.isCallExpression(node) ||
    !ts.isPropertyAccessExpression(node.expression) ||
    node.expression.name.text !== method ||
    node.arguments.length !== expected.length
  )
    return;
  if (
    expected.every((value, index) => {
      const argument = node.arguments[index];
      return typeof value === 'number'
        ? ts.isNumericLiteral(argument) && Number(argument.text) === value
        : ts.isStringLiteralLike(argument) && argument.text === value;
    })
  )
    return node.expression.expression;
}

// Only recognize a backslash plus two hex digits derived from the matched character.
function encodesFilterCharacter(replacement: Expression) {
  if (!ts.isArrowFunction(replacement) && !ts.isFunctionExpression(replacement)) return false;
  if (replacement.modifiers?.length || replacement.asteriskToken || replacement.parameters.length !== 1) return false;
  const [parameter] = replacement.parameters;
  if (!ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return false;
  const body = replacement.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 && body.statements[0];
  const result = statement && ts.isReturnStatement(statement) ? statement.expression : body;
  if (
    !result ||
    !ts.isBinaryExpression(result) ||
    result.operatorToken.kind !== ts.SyntaxKind.PlusToken ||
    !ts.isStringLiteralLike(result.left) ||
    result.left.text !== '\\'
  )
    return false;
  const digits = methodReceiver(result.right, 'padStart', [2, '0']);
  const code = digits && methodReceiver(digits, 'toString', [16]);
  const character = code && methodReceiver(code, 'charCodeAt', [0]);
  return !!character && ts.isIdentifier(character) && character.text === parameter.name.text;
}

function isLdapFilterEscape(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(call.expression);
  if (isLdapEscapeModuleMember(callee, 'filter', checker)) return true;
  if (!ts.isPropertyAccessExpression(callee) || (callee.name.text !== 'replace' && callee.name.text !== 'replaceAll'))
    return false;
  const [pattern, replacement] = call.arguments;
  return Boolean(
    pattern &&
    ts.isRegularExpressionLiteral(pattern) &&
    isRfc4515CharClass(pattern.text) &&
    replacement &&
    ((ts.isStringLiteralLike(replacement) && /^(?:\\[\da-fA-F]{2})*$/.test(replacement.text)) ||
      encodesFilterCharacter(replacement)) &&
    couldBeString(callee.expression, checker),
  );
}

export {
  isNumericCall,
  isNumericFunction,
  isPrunedType,
  isGuarded,
  stringIsSafe,
  couldBeString,
  isRegexEscape,
  isLdapFilterEscape,
  isLdapFilterTag,
};
