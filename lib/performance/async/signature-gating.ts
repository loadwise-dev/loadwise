// Whether the text a JSON.parse reads was checked against a signature or HMAC first, so a failed check stops
// every path to the parse.
import { ts } from '../../shared/analysis/compiler.js';
import { calleeName } from '../analysis/call-syntax.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';
import { forEachInScope } from './function-scope.js';
import type { CallExpression, Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// A call that verifies rather than computes a signature: `verifySignature`, `jwt.verify`, Stripe's
// `constructEvent`, `crypto.timingSafeEqual`, `isValidHmac`. `createHmac(...).update(text)`,
// `logSignature(text)` and `verifyCaptcha(...)` only compute, record or check something else.
const SIGNATURE_VERIFIER =
  /^(?:verify|verify\w*(?:signature|hmac|webhook|signed)\w*|timingSafeEqual|constructEvent\w*|(?:validate|check)\w*(?:signature|hmac)\w*|is\w*(?:signature|hmac)\w*valid\w*|isValid\w*(?:signature|hmac)\w*)$/i;

function isPropertyNameOf(identifier: Identifier): boolean {
  const parent = identifier.parent;
  return (
    (ts.isPropertyAccessExpression(parent) && parent.name === identifier) ||
    (ts.isPropertyAssignment(parent) && parent.name === identifier)
  );
}

// The same binding, not merely the same name: `verifyCaptcha({ text: other })` names a property `text`.
function referencesBinding(root: Node, target: Identifier, checker: CheckerAdapter): boolean {
  const targetSymbol = checker.getSymbolAtLocation(target);
  if (!targetSymbol) return false;
  let found = false;
  forEachInScope(root, (candidate) => {
    if (found || !ts.isIdentifier(candidate) || candidate.text !== target.text || isPropertyNameOf(candidate)) return;
    const symbol = ts.isShorthandPropertyAssignment(candidate.parent)
      ? checker.getShorthandAssignmentValueSymbol(candidate.parent)
      : checker.getSymbolAtLocation(candidate);
    found = symbol === targetSymbol;
  });
  return found;
}

function contains(outer: Node, inner: Node): boolean {
  return inner.pos >= outer.pos && inner.end <= outer.end;
}

function exitsAlways(statement: Node): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  const last = ts.isBlock(statement) ? statement.statements.at(-1) : undefined;
  return last !== undefined && exitsAlways(last);
}

// A verifier whose result says pass or fail does nothing when that result is dropped: `verify(text);`
// as a statement only protects when the verifier throws, so a boolean return does not gate.
function returnsVerdict(call: CallExpression, checker: CheckerAdapter): boolean {
  try {
    const type = checker.getTypeAtLocation(call);
    const settled = checker.getAwaitedType(type) ?? type;
    return (settled.flags & ts.TypeFlags.BooleanLike) !== 0;
  } catch {
    return false;
  }
}

// The statement runs on every path to the parse: it sits directly in a block that also holds the parse,
// so `if (req.user) verify(text);` does not count.
function runsBefore(statement: Node, parse: Node): boolean {
  return contains(statement.parent, parse);
}

type VerifiedBranch = { test: Node; passing: Node | undefined; failing: Node | undefined };

// Which branch of an enclosing `if` or ternary runs only when the verifier passed. Walking up,
// `negated` means "this expression is false implies the verifier passed": `&&` keeps a positive
// operand's guarantee, `||` keeps a negated one's, and anything else breaks the chain.
function verifiedBranch(outer: Node): VerifiedBranch | undefined {
  let negated = false;
  for (let current: Node = outer; ; current = current.parent) {
    const parent = current.parent;
    if (isConditionOf(current)) {
      const [whenTrue, whenFalse] = ts.isIfStatement(parent)
        ? [parent.thenStatement, parent.elseStatement]
        : ts.isConditionalExpression(parent)
          ? [parent.whenTrue, parent.whenFalse]
          : [undefined, undefined];
      return negated
        ? { test: parent, passing: whenFalse, failing: whenTrue }
        : { test: parent, passing: whenTrue, failing: whenFalse };
    }
    if (ts.isParenthesizedExpression(parent)) continue;
    if (ts.isPrefixUnaryExpression(parent) && parent.operator === ts.SyntaxKind.ExclamationToken) {
      negated = !negated;
      continue;
    }
    const keeps = negated ? ts.SyntaxKind.BarBarToken : ts.SyntaxKind.AmpersandAmpersandToken;
    if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === keeps) continue;
    return undefined;
  }
}

// `if (verify(text)) return JSON.parse(text);` or `if (!verify(text)) return null; ... JSON.parse(text)`.
function conditionGuards(outer: Node, parse: Node): boolean {
  const branch = verifiedBranch(outer);
  if (!branch) return false;
  if (branch.passing && contains(branch.passing, parse)) return true;
  return (
    ts.isIfStatement(branch.test) && !!branch.failing && exitsAlways(branch.failing) && runsBefore(branch.test, parse)
  );
}

// A verifier only protects the parse when a failure stops every path to it: the call throws as its own
// statement (awaited or not), or its result decides an `if` or ternary whose passing side holds the parse.
function gatesExecution(call: CallExpression, parse: Node, checker: CheckerAdapter): boolean {
  let outer: Node = call;
  while (ts.isAwaitExpression(outer.parent) || ts.isParenthesizedExpression(outer.parent)) outer = outer.parent;
  if (ts.isExpressionStatement(outer.parent)) return !returnsVerdict(call, checker) && runsBefore(outer.parent, parse);
  if (conditionGuards(outer, parse)) return true;
  // Stripe's `const event = constructEvent(...)` throws on a bad signature, so binding its result gates too.
  const declaration = outer.parent;
  return (
    ts.isVariableDeclaration(declaration) &&
    (calleeName(call) ?? '').startsWith('constructEvent') &&
    ts.isVariableDeclarationList(declaration.parent) &&
    runsBefore(declaration.parent.parent, parse)
  );
}

function isConditionOf(node: Node): boolean {
  const parent = node.parent;
  return (
    (ts.isIfStatement(parent) && parent.expression === node) ||
    (ts.isConditionalExpression(parent) && parent.condition === node)
  );
}

// The text being parsed was passed to a signature or HMAC verifier earlier in the same function, and a
// failed verification stops every path to the parse.
function isSignatureCheckedBefore(node: CallExpression, checker: CheckerAdapter): boolean {
  const text = ts.skipOuterExpressions(node.arguments[0]);
  const owner = enclosingFunction(node);
  if (!ts.isIdentifier(text) || !owner) return false;
  let checked = false;
  forEachInScope(owner, (candidate) => {
    if (checked || !ts.isCallExpression(candidate) || candidate.end > node.pos) return;
    checked =
      SIGNATURE_VERIFIER.test(calleeName(candidate) ?? '') &&
      candidate.arguments.some((argument) => referencesBinding(argument, text, checker)) &&
      gatesExecution(candidate, node, checker);
  });
  return checked;
}

export { isSignatureCheckedBefore };
