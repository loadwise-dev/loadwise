// Transformations that cannot undo a backslash escape already applied to a string. The escape-replace
// rule uses them to keep following the escaped value across a map callback or a conditional rewrite.
import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { declarationsOf, unwrap } from '../exposure/frontend-security.js';
import { isReassigned } from '../taint/guards.js';
import type { BinaryExpression, Block, CallExpression, Expression, Node, ParameterDeclaration } from 'typescript';
import type { SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

const BACKSLASH = '\\';
const KEEPING_METHODS = new Set(['trim', 'trimStart', 'trimEnd']);
const REPLACE_METHODS = new Set(['replace', 'replaceAll']);
const SAFE_ESCAPE_LETTERS = /^[dswbBnrt]$/;
const ESCAPED_PUNCTUATION = /^[^\da-z\\]$/i;
const ALPHANUMERIC = /^[\da-z]$/i;
const LOOKAHEAD_PREFIXES = new Set([':', '=', '!']);

function isSafeRangeDash(source: string, index: number): boolean {
  const before = source[index - 1];
  const after = source[index + 1];
  if (before === '[' || after === ']') return true;
  return ALPHANUMERIC.test(before) && ALPHANUMERIC.test(after) && source[index - 2] !== BACKSLASH;
}

// Regex source that never consumes a backslash: no wildcard, negated class, class escape such as `\D`,
// character-code escape, backreference or range outside letters and digits.
function regexCannotMatchBackslash(source: string): boolean {
  let inClass = false;
  for (let index = 0; index < source.length; index++) {
    const character = source[index];
    if (character === BACKSLASH) {
      const escaped = source[++index];
      if (escaped === undefined || !(SAFE_ESCAPE_LETTERS.test(escaped) || ESCAPED_PUNCTUATION.test(escaped)))
        return false;
    } else if (inClass) {
      if (character === ']') inClass = false;
      else if (character === '^' && source[index - 1] === '[') return false;
      else if (character === '-' && !isSafeRangeDash(source, index)) return false;
    } else if (character === '[') inClass = true;
    else if (character === '.') return false;
    else if (character === '(' && source[index + 1] === '?' && !LOOKAHEAD_PREFIXES.has(source[index + 2])) return false;
  }
  return !inClass;
}

function patternKeepsBackslashes(pattern: Expression): boolean {
  const value = unwrap(pattern);
  if (ts.isStringLiteralLike(value)) return value.text !== '' && !value.text.includes(BACKSLASH);
  if (!ts.isRegularExpressionLiteral(value)) return false;
  const end = value.text.lastIndexOf('/');
  const source = value.text.slice(1, end);
  const flags = value.text.slice(end + 1);
  return !flags.includes('y') && regexCannotMatchBackslash(source) && !canMatchEmpty(source, flags);
}

// An empty match can fall between the two characters of an escaped backslash pair and split it.
function canMatchEmpty(source: string, flags: string): boolean {
  try {
    return new RegExp(source, flags).test('');
  } catch {
    return true;
  }
}

// A backslash in the replacement is only safe when it escapes the character after it; a bare or doubled one
// can pair up with the escape applied later.
function replacementAddsBareBackslash(replacement: string): boolean {
  return replacement.replaceAll(/\\[^\\]/g, '').includes(BACKSLASH);
}

function isStringMethodName(nameNode: Node, context: SecurityRuleContext): boolean {
  const declarations = declarationsOf(nameNode, context);
  return (
    declarations.length > 0 &&
    declarations.every(
      (declaration) =>
        isDefaultLibrary(context.checker, declaration.getSourceFile()) &&
        ts.isInterfaceDeclaration(declaration.parent) &&
        declaration.parent.name.text === 'String',
    )
  );
}

function isKeepingCall(call: CallExpression, name: string): boolean {
  if (KEEPING_METHODS.has(name)) return true;
  if (!REPLACE_METHODS.has(name) || call.arguments.length !== 2) return false;
  const replacement = unwrap(call.arguments[1]);
  return (
    ts.isStringLiteralLike(replacement) &&
    !replacementAddsBareBackslash(replacement.text) &&
    patternKeepsBackslashes(call.arguments[0])
  );
}

function sliceOfRoot(
  expression: Expression,
  root: SymbolAdapter,
  argumentCount: number,
  context: SecurityRuleContext,
): CallExpression | undefined {
  const value = unwrap(expression);
  if (!ts.isCallExpression(value) || value.arguments.length !== argumentCount) return;
  const callee = unwrap(value.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'slice') return;
  const receiver = unwrap(callee.expression);
  const isRoot = ts.isIdentifier(receiver) && context.checker.getSymbolAtLocation(receiver) === root;
  return isRoot && isStringMethodName(callee.name, context) ? value : undefined;
}

// `value.replace(...)` layers around `inner`, each one keeping backslashes.
function peelKeepingReplaces(expression: Expression, context: SecurityRuleContext): Expression | undefined {
  let current = unwrap(expression);
  while (ts.isCallExpression(current)) {
    const callee = unwrap(current.expression);
    if (!ts.isPropertyAccessExpression(callee) || !REPLACE_METHODS.has(callee.name.text)) return current;
    if (!isKeepingCall(current, callee.name.text) || !isStringMethodName(callee.name, context)) return;
    current = unwrap(callee.expression);
  }
  return current;
}

// `value.slice(0, k) + value.slice(k)`: the two halves together hold every character exactly once, so no
// backslash pair is split or dropped.
function isSlicePartition(binary: BinaryExpression, root: SymbolAdapter, context: SecurityRuleContext): boolean {
  const leftCore = peelKeepingReplaces(binary.left, context);
  const prefix = leftCore && sliceOfRoot(leftCore, root, 2, context);
  const suffix = sliceOfRoot(binary.right, root, 1, context);
  if (!prefix || !suffix) return false;
  const [start, split] = prefix.arguments.map((argument) => unwrap(argument));
  const [suffixStart] = suffix.arguments.map((argument) => unwrap(argument));
  if (!ts.isNumericLiteral(start) || start.text !== '0' || !ts.isIdentifier(split) || !ts.isIdentifier(suffixStart))
    return false;
  const symbol = context.checker.getSymbolAtLocation(split);
  return !!symbol && symbol === context.checker.getSymbolAtLocation(suffixStart);
}

// Whether `expression` is `root` with only trimming, a slice partition, concatenated backslash-free text or
// replacements of text that is not a backslash applied to it.
function keepsBackslashes(expression: Expression, root: SymbolAdapter, context: SecurityRuleContext): boolean {
  const value = unwrap(expression);
  if (ts.isIdentifier(value)) return context.checker.getSymbolAtLocation(value) === root;
  if (ts.isStringLiteralLike(value)) return !value.text.includes(BACKSLASH);
  if (ts.isBinaryExpression(value)) {
    if (value.operatorToken.kind === ts.SyntaxKind.PlusToken && isSlicePartition(value, root, context)) return true;
    return (
      value.operatorToken.kind === ts.SyntaxKind.PlusToken &&
      keepsBackslashes(value.left, root, context) &&
      keepsBackslashes(value.right, root, context)
    );
  }
  if (!ts.isCallExpression(value)) return false;
  const callee = unwrap(value.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  return (
    isKeepingCall(value, callee.name.text) &&
    isStringMethodName(callee.name, context) &&
    keepsBackslashes(callee.expression, root, context)
  );
}

function returnedExpressions(body: Node): (Expression | undefined)[] {
  const returned: (Expression | undefined)[] = [];
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) returned.push(node.expression);
    ts.forEachChild(node, visit);
  })(body);
  return returned;
}

function endsWithReturn(body: Block): boolean {
  const last = body.statements[body.statements.length - 1];
  return !!last && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

// A map callback whose every result is its element with only backslash-keeping edits.
function returnsKeptElement(callback: Expression | undefined, context: SecurityRuleContext): boolean {
  const mapper = callback && unwrap(callback);
  if (!mapper || (!ts.isArrowFunction(mapper) && !ts.isFunctionExpression(mapper))) return false;
  if (mapper.modifiers?.some(({ kind }) => kind === ts.SyntaxKind.AsyncKeyword)) return false;
  if (ts.isFunctionExpression(mapper) && mapper.asteriskToken) return false;
  const [element] = mapper.parameters;
  const isPlain = (parameter: ParameterDeclaration) =>
    ts.isIdentifier(parameter.name) && !parameter.dotDotDotToken && !parameter.initializer;
  if (!element || !mapper.parameters.every(isPlain) || !ts.isIdentifier(element.name)) return false;
  const symbol = context.checker.getSymbolAtLocation(element.name);
  if (!symbol || isReassigned(mapper.body, symbol, context.checker)) return false;
  if (ts.isBlock(mapper.body) && !endsWithReturn(mapper.body)) return false;
  const results = ts.isBlock(mapper.body) ? returnedExpressions(mapper.body) : [mapper.body];
  return results.length > 0 && results.every((result) => !!result && keepsBackslashes(result, symbol, context));
}

function isOtherWrite(node: Node, symbol: SymbolAdapter, context: SecurityRuleContext): boolean {
  if (ts.isIdentifier(node) && node.text === symbol.name && ts.isAssignmentTarget(node)) {
    return context.checker.getSymbolAtLocation(node) === symbol;
  }
  const isUnaryWrite =
    (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken);
  return isUnaryWrite && isReassigned(node, symbol, context.checker);
}

function isKeptAssignment(node: Node, symbol: SymbolAdapter, context: SecurityRuleContext): boolean {
  if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const target = unwrap(node.left);
  return (
    ts.isIdentifier(target) &&
    context.checker.getSymbolAtLocation(target) === symbol &&
    keepsBackslashes(node.right, symbol, context)
  );
}

// A conditional statement whose only writes to the variable are backslash-keeping edits of its own value.
function onlyKeepsBackslashes(statement: Node, symbol: SymbolAdapter, context: SecurityRuleContext): boolean {
  if (!ts.isIfStatement(statement)) return false;
  return (function visit(node: Node): boolean {
    if (ts.isFunctionLike(node)) return !isReassigned(node, symbol, context.checker);
    if (isKeptAssignment(node, symbol, context)) return true;
    if (isOtherWrite(node, symbol, context)) return false;
    return !ts.forEachChild(node, (child) => (visit(child) ? undefined : true));
  })(statement);
}

export { onlyKeepsBackslashes, returnsKeptElement };
