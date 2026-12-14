// Math.random() output that ends up as a token, code or secret.
import { ts } from '../../shared/analysis/compiler.js';
import {
  isUnshadowedGlobal,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { propertyKeyName, lastSegment, nameWords, functionName, referencesOf } from './shared.js';
import type { CallExpression, Expression, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';

const secretSubstrings = /token|secret|password|passwd|nonce|session|apiKey|resetCode|verif|invite|coupon|csrf/i;
// Short words that appear inside unrelated names (`mapping`, `footprint`, `asalt`), so they must be
// whole words.
const secretWords = new Set(['pin', 'otp', 'salt']);
const harmlessName = /jitter|delay|backoff|retry|sample|shuffle|color|index|offset|percent/i;
const identifierName = /^id$|[a-z0-9]Id$/;
const valueCarryingMathFunctions = new Set(['floor', 'round', 'ceil', 'trunc', 'abs']);
const valueCarryingConversions = new Set(['String', 'Number', 'parseInt', 'parseFloat', 'BigInt']);
const valueCarryingStringMethods = new Set([
  'toString',
  'substring',
  'substr',
  'slice',
  'toFixed',
  'toUpperCase',
  'toLowerCase',
  'padStart',
  'padEnd',
  'replace',
  'concat',
]);
const carryingOperators = () =>
  new Set([
    ts.SyntaxKind.PlusToken,
    ts.SyntaxKind.MinusToken,
    ts.SyntaxKind.AsteriskToken,
    ts.SyntaxKind.SlashToken,
    ts.SyntaxKind.PercentToken,
    ts.SyntaxKind.AsteriskAsteriskToken,
    ts.SyntaxKind.BarBarToken,
    ts.SyntaxKind.QuestionQuestionToken,
  ]);
const followDepthLimit = 2;
const aliasDepthLimit = 4;
const message =
  '`Math.random()` is predictable and must not produce tokens, codes or secrets. Use `crypto.randomBytes`, `crypto.randomInt` or `crypto.randomUUID`.';

function isConstDeclaration(declaration: VariableDeclaration) {
  return (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
}

// `Math.random`, `Math['random']`, `const { random } = Math` and `const pick = Math.random`, with
// the global `Math`.
function isMathRandom(callee: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(callee);
  if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))
    return (
      staticMemberName(value) === 'random' && isUnshadowedGlobal(unwrapExpression(value.expression), 'Math', checker)
    );
  if (!ts.isIdentifier(value) || depth >= aliasDepthLimit) return false;
  const symbol = checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (declaration && ts.isVariableDeclaration(declaration))
    return (
      isConstDeclaration(declaration) &&
      !!declaration.initializer &&
      isMathRandom(declaration.initializer, checker, depth + 1)
    );
  if (
    !declaration ||
    !ts.isBindingElement(declaration) ||
    declaration.dotDotDotToken ||
    !ts.isObjectBindingPattern(declaration.parent)
  )
    return false;
  const variable = declaration.parent.parent;
  if (!ts.isVariableDeclaration(variable) || !isConstDeclaration(variable) || !variable.initializer) return false;
  const member = declaration.propertyName
    ? staticPropertyName(declaration.propertyName)
    : ts.isIdentifier(declaration.name)
      ? declaration.name.text
      : undefined;
  return member === 'random' && isUnshadowedGlobal(unwrapExpression(variable.initializer), 'Math', checker);
}

function classifyName(name: string | undefined) {
  if (!name || harmlessName.test(name)) return;
  if (secretSubstrings.test(name) || nameWords(name).some((word) => secretWords.has(word))) return 'secret';
  if (identifierName.test(name)) return 'identifier';
}

function valueCarryingParent(current: Node): Node | undefined {
  const parent = current.parent;
  if (
    (ts.isOuterExpression(parent) && parent.expression === current) ||
    (ts.isConditionalExpression(parent) && parent.condition !== current) ||
    ts.isTemplateSpan(parent) ||
    ts.isTemplateExpression(parent)
  )
    return parent;
  if (ts.isBinaryExpression(parent) && carryingOperators().has(parent.operatorToken.kind)) return parent;
  if (ts.isElementAccessExpression(parent) && parent.argumentExpression === current) return parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === current) {
    const call = parent.parent;
    if (ts.isCallExpression(call) && call.expression === parent && valueCarryingStringMethods.has(parent.name.text))
      return call;
  }
  if (ts.isCallExpression(parent) && parent.arguments.some((argument) => argument === current)) {
    const callee = ts.skipOuterExpressions(parent.expression);
    if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'charAt' && parent.arguments[0] === current)
      return parent;
    const carries = ts.isPropertyAccessExpression(callee)
      ? ts.isIdentifier(callee.expression) &&
        callee.expression.text === 'Math' &&
        valueCarryingMathFunctions.has(callee.name.text)
      : ts.isIdentifier(callee) && valueCarryingConversions.has(callee.text);
    if (carries) return parent;
  }
}

// Chase only a bounded number of local aliases; terminal assignments and returns need no reference
// search.
function landingNames(start: Node, context: SecurityRuleContext, depth = 0): (string | undefined)[] {
  let current = start;
  for (let next: Node | undefined; current.parent && (next = valueCarryingParent(current));) current = next;
  const parent = current.parent;
  if (!parent) return [];
  if (
    ts.isBinaryExpression(parent) &&
    (parent.operatorToken.kind === ts.SyntaxKind.EqualsToken ||
      parent.operatorToken.kind === ts.SyntaxKind.PlusEqualsToken) &&
    parent.right === current
  )
    return [lastSegment(parent.left)];
  if (ts.isPropertyAssignment(parent) || ts.isPropertyDeclaration(parent)) return [propertyKeyName(parent.name)];
  if (ts.isParameter(parent) && parent.initializer === current)
    return ts.isIdentifier(parent.name) ? [parent.name.text] : [];
  if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)) {
    const names: (string | undefined)[] = [parent.name.text];
    if (depth < followDepthLimit) {
      const scope = enclosingFunction(parent) ?? context.sourceFile;
      for (const reference of referencesOf(parent.name, scope, context.checker))
        names.push(...landingNames(reference, context, depth + 1));
    }
    return names;
  }
  if (ts.isReturnStatement(parent)) {
    const fn = enclosingFunction(parent);
    return fn ? [functionName(fn)] : [];
  }
  if (ts.isArrowFunction(parent) && parent.body === current) return [functionName(parent)];
  return [];
}

// `Math.random() < 0.5 ? 'alpha' : 'beta'`: the test picks one of two literals, so the result is
// one of two values anyone can read in the source.
function literalChoice(call: CallExpression) {
  let current: Node = call;
  for (;;) {
    const parent = current.parent;
    const isNegation = ts.isPrefixUnaryExpression(parent) && parent.operator === ts.SyntaxKind.ExclamationToken;
    if (!ts.isOuterExpression(parent) && !ts.isBinaryExpression(parent) && !isNegation) break;
    current = parent;
  }
  const choice = current.parent;
  if (!ts.isConditionalExpression(choice) || choice.condition !== current) return;
  const isLiteral = (branch: Expression) => {
    const value = ts.skipOuterExpressions(branch);
    return ts.isStringLiteralLike(value) || ts.isNumericLiteral(value);
  };
  return isLiteral(choice.whenTrue) && isLiteral(choice.whenFalse) ? choice : undefined;
}

function checkLiteralChoice(call: CallExpression, context: SecurityRuleContext) {
  const choice = literalChoice(call);
  if (choice && landingNames(choice, context).map(classifyName).includes('secret'))
    context.report(
      call,
      'insecure-random-for-secret',
      message,
      'The value only picks between fixed literals; confirm neither one is used as a secret.',
    );
}

function checkMathRandom(call: CallExpression, context: SecurityRuleContext) {
  if (!isMathRandom(call.expression, context.checker)) return;
  const names = landingNames(call, context);
  if (names.length === 0) return checkLiteralChoice(call, context);
  if (names[0] && /(?:MessageId|CorrelationId)$/i.test(names[0])) {
    return context.report(
      call,
      'insecure-random-for-secret',
      message,
      'The value is only used as a message or correlation identifier; confirm it is not a secret or capability.',
    );
  }
  const classes = names.map(classifyName);
  if (classes.includes('secret')) return context.report(call, 'insecure-random-for-secret', message);
  if (classes.includes('identifier'))
    context.report(
      call,
      'insecure-random-for-secret',
      message,
      'The value is only used as an identifier; confirm it is not a secret or capability.',
    );
}

export { checkMathRandom, landingNames, classifyName, message as mathRandomMessage };
