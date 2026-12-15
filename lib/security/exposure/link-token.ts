import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { isProjectFunction, returnStatements } from '../../shared/analysis/function-syntax.js';
import { importedFrom } from '../bindings.js';
import { resolveConstant } from '../auth-crypto/shared.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { methodName, unwrapAwaited } from './literals.js';
import type { CallExpression, Identifier, Node, Block, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

function soleUse(name: Identifier, body: Node, checker: CheckerAdapter) {
  const uses = referencesOf(name, body, checker).filter(
    ({ parent }) =>
      !(
        ts.isPrefixUnaryExpression(parent) &&
        parent.operator === ts.SyntaxKind.ExclamationToken &&
        ts.isIfStatement(parent.parent)
      ),
  );
  return uses.length === 1 ? uses[0] : undefined;
}

// Follow only direct, unambiguous argument bindings. Forwarding the token for
// another use as well could make it a general credential.
function forwardedUse(use: Identifier, checker: CheckerAdapter) {
  const object = ts.isShorthandPropertyAssignment(use.parent) ? use.parent.parent : undefined;
  const argument = object ?? use;
  const call = argument.parent;
  if (!ts.isCallExpression(call) || call.arguments.some((argument) => ts.isSpreadElement(argument))) return;
  const method = checker.getResolvedSignature(call)?.declaration;
  if (!method || !ts.isMethodDeclaration(method) || !method.body) return;
  const parameter = method.parameters[call.arguments.indexOf(argument)]?.name;
  if (!parameter) return;
  if (!object) return ts.isIdentifier(parameter) ? soleUse(parameter, method.body, checker) : undefined;
  if (!ts.isObjectBindingPattern(parameter) || object.properties.some((property) => ts.isSpreadAssignment(property)))
    return;
  const binding = parameter.elements.find(
    ({ propertyName, name }) => !propertyName && ts.isIdentifier(name) && name.text === use.text,
  );
  return binding && ts.isIdentifier(binding.name) ? soleUse(binding.name, method.body, checker) : undefined;
}

function resultOf(call: CallExpression, scope: 'route' | 'verifier') {
  const value = ts.isAwaitExpression(call.parent) ? call.parent : call;
  const result = value.parent;
  if (!ts.isVariableDeclaration(result) || !ts.isIdentifier(result.name) || !isConstDeclaration(result)) return;
  const statement = result.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return;
  const next = statement.parent.statements[statement.parent.statements.indexOf(statement) + 1];
  if (!next || !ts.isIfStatement(next)) return;
  const exit = ts.isBlock(next.thenStatement) ? next.thenStatement.statements.at(-1) : next.thenStatement;
  if (!exit || (!ts.isThrowStatement(exit) && !(scope === 'route' && ts.isReturnStatement(exit) && !exit.expression)))
    return;
  return { name: result.name, condition: next.expression };
}

function rejectsMismatch(
  condition: Expression,
  name: Identifier,
  checker: CheckerAdapter,
  matches: (field: string, expected: Expression) => boolean,
): boolean {
  if (!ts.isBinaryExpression(condition)) return false;
  if (condition.operatorToken.kind === ts.SyntaxKind.BarBarToken)
    return (
      rejectsMismatch(condition.left, name, checker, matches) ||
      rejectsMismatch(condition.right, name, checker, matches)
    );
  const { left, right } = condition;
  return (
    condition.operatorToken.kind === ts.SyntaxKind.ExclamationEqualsEqualsToken &&
    ts.isPropertyAccessExpression(left) &&
    checker.getSymbolAtLocation(left.expression)?.valueDeclaration === name.parent &&
    matches(left.name.text, right)
  );
}

// A redirect token indexes a server-side record. Require the same cache
// and key factory on issuance, with an explicit expiry on the write.
function expiringLookup(call: CallExpression, checker: CheckerAdapter) {
  const reader = checker.getResolvedSignature(call)?.declaration;
  if (!reader || !ts.isMethodDeclaration(reader) || !reader.body || reader.body.statements.length !== 1) return false;
  const statement = reader.body.statements[0];
  const get = ts.isReturnStatement(statement) && unwrapAwaited(statement.expression);
  if (!get || !ts.isCallExpression(get) || !ts.isPropertyAccessExpression(get.expression) || methodName(get) !== 'get')
    return false;
  const key = get.arguments[0];
  if (
    !key ||
    !ts.isCallExpression(key) ||
    !key.arguments[0] ||
    !reader.parameters[0] ||
    checker.getSymbolAtLocation(key.arguments[0])?.valueDeclaration !== reader.parameters[0]
  )
    return false;
  const cache = checker.getSymbolAtLocation(get.expression.expression);
  const factory = checker.getResolvedSignature(key)?.declaration;
  if (!cache || !factory || !ts.isClassDeclaration(reader.parent)) return false;
  let found = false;
  function missingLifetime(node: Node): boolean {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      methodName(node) === 'set' &&
      checker.getSymbolAtLocation(node.expression.expression) === cache
    ) {
      const [written, , ttl] = node.arguments;
      if (written && ts.isCallExpression(written) && checker.getResolvedSignature(written)?.declaration === factory) {
        found = true;
        if (!hasLifetime(node, ttl, checker)) return true;
      }
    }
    return ts.forEachChild(node, missingLifetime) ?? false;
  }
  return !missingLifetime(reader.parent) && found;
}

const lifetimeName = /(?:ttl|max_?age|_age|expiry|expires_?in)$/i;

function positiveLifetime(expression: Expression, checker: CheckerAdapter): boolean {
  const value = resolveConstant(expression, checker);
  if (ts.isNumericLiteral(value)) return Number.isFinite(Number(value.text)) && Number(value.text) > 0;
  return (
    ts.isIdentifier(value) &&
    lifetimeName.test(value.text) &&
    !!checker.getSymbolAtLocation(value)?.declarations?.some(ts.isImportSpecifier)
  );
}

function hasLifetime(set: CallExpression, ttl: Expression | undefined, checker: CheckerAdapter) {
  if (!ttl) return false;
  // A resolved two-argument Map.set ignores a third value. For packages
  // without declarations, require an explicit imported lifetime instead.
  const signature = checker.getResolvedSignature(set)?.declaration;
  if (signature) {
    if (!ts.isMethodDeclaration(signature) && !ts.isMethodSignature(signature)) return false;
    const parameter = signature.parameters[2]?.name;
    if (!parameter || !ts.isIdentifier(parameter) || !lifetimeName.test(parameter.text)) return false;
    const value = resolveConstant(ttl, checker);
    if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.AsteriskToken)
      return positiveLifetime(value.left, checker) && positiveLifetime(value.right, checker);
    return positiveLifetime(value, checker);
  }
  return (
    ts.isIdentifier(ttl) &&
    lifetimeName.test(ttl.text) &&
    checker.getSymbolAtLocation(ttl)?.declarations?.some(ts.isImportSpecifier)
  );
}

function scopedRedirect(use: Identifier, request: Identifier, checker: CheckerAdapter) {
  const call = use.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== use || call.arguments.length !== 1) return false;
  const result = resultOf(call, 'route');
  return (
    !!result &&
    rejectsMismatch(
      result.condition,
      result.name,
      checker,
      (field, expected) =>
        /id$/i.test(field) &&
        ts.isPropertyAccessExpression(expected) &&
        ts.isPropertyAccessExpression(expected.expression) &&
        expected.expression.name.text === 'params' &&
        checker.getSymbolAtLocation(expected.expression.expression) === checker.getSymbolAtLocation(request),
    ) &&
    expiringLookup(call, checker)
  );
}

function jwtVerification(call: CallExpression, checker: CheckerAdapter): boolean {
  if (call.arguments.length < 2 || call.arguments.some((argument) => ts.isSpreadElement(argument))) return false;
  const callee = call.expression;
  if (ts.isPropertyAccessExpression(callee) && callee.name.text === 'verify') {
    const source = importedFrom(callee.expression, checker);
    return source?.module === 'jsonwebtoken' && (source.exported === '*' || source.exported === 'default');
  }
  const source = importedFrom(callee, checker);
  return source?.module === 'jsonwebtoken' && source.exported === 'verify';
}

// A wrapper may choose different signing keys, but every return path must
// supply claims verified from the same token, including fallback paths.
function returnsVerifiedClaims(call: CallExpression, checker: CheckerAdapter): boolean {
  if (jwtVerification(call, checker)) return true;
  const target = checker.getResolvedSignature(call)?.declaration;
  if (!isProjectFunction(target)) return false;
  const token = target.parameters[0];
  if (!token || !ts.isIdentifier(token.name) || token.dotDotDotToken || token.initializer) return false;
  if (referencesOf(token.name, target.body, checker).some((use) => ts.isAssignmentTarget(use))) return false;
  const returns = returnStatements(target);
  return (
    returns.length > 0 &&
    returns.every(({ expression }) => {
      const value = unwrapAwaited(expression);
      if (value && ts.isIdentifier(value)) {
        const binding = checker.getSymbolAtLocation(value)?.valueDeclaration;
        if (!binding || !ts.isVariableDeclaration(binding) || !ts.isIdentifier(binding.name)) return false;
        const reads = referencesOf(binding.name, target.body, checker);
        if (reads.length !== 1 || reads[0] !== value) return false;
      }
      const verification = value && ts.isIdentifier(value) ? constInitializer(value, checker) : value;
      if (!verification || !ts.isCallExpression(verification) || !jwtVerification(verification, checker)) return false;
      return checker.getSymbolAtLocation(verification.arguments[0])?.valueDeclaration === token;
    })
  );
}

function scopedDownload(use: Identifier, checker: CheckerAdapter) {
  const service = forwardedUse(use, checker);
  const verifier = service && forwardedUse(service, checker);
  const call = verifier?.parent;
  if (!call || !ts.isCallExpression(call) || call.arguments[0] !== verifier || !returnsVerifiedClaims(call, checker))
    return false;
  const result = resultOf(call, 'verifier');
  if (!result) return false;
  const verifierMethod = ts.findAncestor(call, ts.isMethodDeclaration);
  if (!verifierMethod) return false;
  return (
    rejectsMismatch(
      result.condition,
      result.name,
      checker,
      (field, expected) =>
        /id$/i.test(field) &&
        ts.isIdentifier(expected) &&
        verifierMethod.parameters.some(
          (parameter) => parameter === checker.getSymbolAtLocation(expected)?.valueDeclaration,
        ),
    ) &&
    rejectsMismatch(
      result.condition,
      result.name,
      checker,
      (field, expected) =>
        field === 'purpose' &&
        ts.isStringLiteralLike(expected) &&
        /(?:^|[-_])(download|export|attachment)(?:$|[-_])/i.test(expected.text),
    )
  );
}

export function hasScopedLinkToken(
  node: Node,
  body: Block,
  action: 'redirect' | 'download',
  checker: CheckerAdapter,
): boolean {
  if (action === 'download' && ts.isDecorator(node.parent) && ts.isParameter(node.parent.parent)) {
    const name = node.parent.parent.name;
    const use = ts.isIdentifier(name) && soleUse(name, body, checker);
    return !!use && scopedDownload(use, checker);
  }
  if (
    action !== 'redirect' ||
    !ts.isPropertyAccessExpression(node) ||
    !ts.isPropertyAccessExpression(node.expression) ||
    !ts.isIdentifier(node.expression.expression)
  )
    return false;
  // Both reads in a typeof guard refer to the same query member.
  const parent = ts.isTypeOfExpression(node.parent) ? node.parent.parent.parent : node.parent;
  if (
    !ts.isConditionalExpression(parent) ||
    !ts.isBinaryExpression(parent.condition) ||
    parent.condition.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken ||
    !ts.isStringLiteral(parent.condition.right) ||
    parent.condition.right.text !== 'string' ||
    !ts.isTypeOfExpression(parent.condition.left) ||
    parent.condition.left.expression.getText() !== node.getText() ||
    parent.whenTrue.getText() !== node.getText() ||
    !ts.isIdentifier(parent.whenFalse) ||
    parent.whenFalse.text !== 'undefined'
  )
    return false;
  const declaration = parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name) || !isConstDeclaration(declaration))
    return false;
  const use = soleUse(declaration.name, body, checker);
  return !!use && scopedRedirect(use, node.expression.expression, checker);
}
