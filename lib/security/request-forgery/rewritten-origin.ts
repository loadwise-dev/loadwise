import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag, isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  referencesOf,
  staticMemberName,
} from '../../shared/analysis/ast-semantics.js';
import { isGuardedByCondition } from '../taint/guards.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { strip, scopeOf, urlReferenceEscapes } from './shared.js';
import type {
  CallExpression,
  Expression,
  Statement,
  VariableDeclaration,
  Identifier,
  Node,
  NewExpression,
  ParameterDeclaration,
  PropertyAccessExpression,
  ElementAccessExpression,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

const originFields = new Set(['protocol', 'host', 'hostname', 'port']);

function unwrappedUrlIdentifier(expression: Expression, context: SecurityRuleContext): Identifier | undefined {
  let current = strip(expression);
  if (
    ts.isCallExpression(current) &&
    ts.isPropertyAccessExpression(current.expression) &&
    current.expression.name.text === 'toString' &&
    current.arguments.length === 0
  ) {
    current = strip(current.expression.expression);
  } else if (ts.isPropertyAccessExpression(current) && current.name.text === 'href') {
    current = strip(current.expression);
  } else if (ts.isCallExpression(current) && current.arguments.length === 1) {
    const callee = strip(current.expression);
    if (ts.isIdentifier(callee) && callee.text === 'String' && isGlobalIdentifier(callee, context.checker)) {
      current = strip(current.arguments[0]);
    }
  }
  return ts.isIdentifier(current) ? current : undefined;
}

// `url.host` or `url['host']` (any member access) on the tracked `URL` binding itself.
function isMemberOf(
  node: Node,
  symbol: SymbolAdapter,
  context: SecurityRuleContext,
): node is PropertyAccessExpression | ElementAccessExpression {
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return false;
  const receiver = strip(node.expression);
  return ts.isIdentifier(receiver) && context.checker.getSymbolAtLocation(receiver) === symbol;
}

function assignsToUrl(call: CallExpression, symbol: SymbolAdapter, context: SecurityRuleContext): boolean {
  const callee = strip(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  if (staticMemberName(callee) !== 'assign' || !isUnshadowedGlobal(strip(callee.expression), 'Object', context.checker))
    return false;
  const target = strip(call.arguments[0]);
  return call.arguments.length > 1 && ts.isIdentifier(target) && context.checker.getSymbolAtLocation(target) === symbol;
}

// The router supplies an HTTP Request to server loaders and actions. A Request annotation
// alone does not prove this, since a caller can construct a Request with another scheme.
function routeRequestParameter(parameter: ParameterDeclaration): boolean {
  const handler = parameter.parent;
  if (!ts.isFunctionDeclaration(handler) || handler.parameters[0] !== parameter || parameter.initializer) return false;
  if (!hasBitFlag(ts.getCombinedModifierFlags(handler), ts.ModifierFlags.Export)) return false;
  if (!parameter.type || !ts.isTypeReferenceNode(parameter.type)) return false;
  const name = parameter.type.typeName;
  const type = ts.isIdentifier(name) ? name.text : name.right.text;
  return (
    (handler.name?.text === 'loader' && /^Loader(?:Function)?Args$/.test(type)) ||
    (handler.name?.text === 'action' && /^Action(?:Function)?Args$/.test(type))
  );
}

function routeRequest(argument: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(argument)) return false;
  const binding = checker.getSymbolAtLocation(argument)?.valueDeclaration;
  if (!binding || !ts.isBindingElement(binding) || binding.initializer || binding.dotDotDotToken) return false;
  const field = binding.propertyName ?? binding.name;
  const parameter = binding.parent.parent;
  if (!ts.isIdentifier(field) || field.text !== 'request' || !ts.isParameter(parameter)) return false;
  if (!routeRequestParameter(parameter) || !ts.isIdentifier(binding.name)) return false;
  const references = referencesOf(binding.name, parameter.parent, checker);
  return references.length === 1 && references[0] === argument;
}

function fromRouteRequest(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isPropertyAccessExpression(input) || input.name.text !== 'url') return false;
  const receiver = input.expression;
  if (routeRequest(receiver, checker)) return true;
  if (!ts.isIdentifier(receiver)) return false;
  const parameter = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !ts.isIdentifier(parameter.name)) return false;
  const helper = parameter.parent;
  if (!ts.isArrowFunction(helper) || helper.parameters[0] !== parameter) return false;
  const reads = referencesOf(parameter.name, helper, checker);
  if (
    reads[0] !== receiver ||
    !reads.every((read) => ts.isPropertyAccessExpression(read.parent) && read.parent.expression === read)
  )
    return false;
  const declaration = helper.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  if (hasBitFlag(ts.getCombinedModifierFlags(declaration), ts.ModifierFlags.Export)) return false;
  const uses = referencesOf(declaration.name, declaration.getSourceFile(), checker);
  return (
    uses.length > 0 &&
    uses.every((use) => {
      const call = use.parent;
      return (
        ts.isCallExpression(call) &&
        call.expression === use &&
        !!call.arguments.length &&
        routeRequest(call.arguments[0], checker)
      );
    })
  );
}

function routeUrlInput(input: Expression, context: SecurityRuleContext): boolean {
  const { checker } = context;
  if (!ts.isIdentifier(input)) return fromRouteRequest(input, checker);
  const original = constInitializer(input, checker);
  if (!original || !ts.isNewExpression(original) || !isUrlConstructor(strip(original.expression), checker))
    return false;
  const source = original.arguments?.[0];
  if (!source || !fromRouteRequest(source, checker) || urlReferenceEscapes(input, input, checker)) return false;
  const symbol = checker.getSymbolAtLocation(input);
  return !!symbol && !hasTaintedOriginWrite(scopeOf(input), symbol, context);
}

// Setting the protocol cannot turn a non-special URL into an HTTP URL. An arbitrary input
// can also override a constructor's fixed base, so only the first argument or a guard proves it.
function hasHttpScheme(
  initializer: NewExpression,
  call: CallExpression,
  symbol: SymbolAdapter,
  context: SecurityRuleContext,
) {
  const input = strip(initializer.arguments?.[0]);
  if (input && (ts.isStringLiteralLike(input) || ts.isTemplateExpression(input))) {
    const prefix = ts.isTemplateExpression(input) ? input.head.text : input.text;
    if (/^https?:/i.test(prefix)) return true;
  }
  if (input && routeUrlInput(input, context)) return true;
  return isGuardedByCondition(call, (condition, truth) => {
    const expected = truth ? ts.SyntaxKind.EqualsEqualsEqualsToken : ts.SyntaxKind.ExclamationEqualsEqualsToken;
    if (!ts.isBinaryExpression(condition) || condition.operatorToken.kind !== expected) return false;
    const left = strip(condition.left);
    const right = strip(condition.right);
    return (
      isMemberOf(left, symbol, context) &&
      staticMemberName(left) === 'protocol' &&
      ts.isStringLiteralLike(right) &&
      (right.text === 'https:' || right.text === 'http:')
    );
  });
}

function hasTaintedOriginWrite(scope: Node, symbol: SymbolAdapter, context: SecurityRuleContext): boolean {
  let tainted = false;
  (function visit(node: Node): void {
    if (tainted) return;
    if (ts.isCallExpression(node) && assignsToUrl(node, symbol, context)) {
      tainted = true;
      return;
    }
    if (
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
      node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
    ) {
      const left = strip(node.left);
      if (isMemberOf(left, symbol, context)) {
        const field = staticMemberName(left);
        // `url[key] = â€¦` may name any origin field, so an unknown key keeps the finding.
        if (field === undefined && ts.isElementAccessExpression(left)) {
          tainted = true;
          return;
        }
        if (
          field !== undefined &&
          (field === 'href' ||
            (originFields.has(field) &&
              (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken || context.taint.trace(node.right, 'url'))))
        ) {
          tainted = true;
          return;
        }
      }
    }
    ts.forEachChild(node, visit);
  })(scope);
  return tainted;
}

function originAssignment(statement: Statement, symbol: SymbolAdapter, context: SecurityRuleContext) {
  if (!ts.isExpressionStatement(statement)) return;
  const assignment = strip(statement.expression);
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const left = strip(assignment.left);
  if (!isMemberOf(left, symbol, context)) return;
  const field = staticMemberName(left);
  if (field && originFields.has(field)) return { field, value: strip(assignment.right) };
}

// Setting host without an explicit port preserves the previous port.
function includesPort(value: Expression) {
  return (
    ts.isStringLiteralLike(value) &&
    /^(?:[\w.-]+|\[[\da-f:]+\]):\d+$/i.test(value.text) &&
    URL.canParse('https://' + value.text)
  );
}

function rewritesOrigin(
  declaration: VariableDeclaration,
  call: CallExpression,
  symbol: SymbolAdapter,
  context: SecurityRuleContext,
) {
  const block = declaration.parent.parent.parent;
  if (!ts.isBlock(block) || call.pos < declaration.end || call.end > block.end) return false;
  const written = new Set<string>();
  for (const statement of block.statements) {
    if (statement.pos < declaration.end) continue;
    if (statement.pos >= call.pos) break;
    const assignment = originAssignment(statement, symbol, context);
    if (!assignment) continue;
    written.add(assignment.field);
    if (assignment.field === 'host' && includesPort(assignment.value)) written.add('port');
  }
  return written.has('protocol') && written.has('port') && (written.has('host') || written.has('hostname'));
}

export function hasFixedRewrittenOrigin(
  call: CallExpression,
  expression: Expression,
  context: SecurityRuleContext,
): boolean {
  const target = unwrappedUrlIdentifier(expression, context);
  if (!target) return false;
  const symbol = context.checker.getSymbolAtLocation(target);
  const declaration = symbol?.valueDeclaration;
  if (
    !symbol ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
  )
    return false;
  const initializer = declaration.initializer && strip(declaration.initializer);
  if (
    !initializer ||
    !ts.isNewExpression(initializer) ||
    !isUrlConstructor(strip(initializer.expression), context.checker)
  )
    return false;
  if (declaration.getSourceFile() !== call.getSourceFile()) return false;
  if (!hasHttpScheme(initializer, call, symbol, context)) return false;
  if (hasTaintedOriginWrite(scopeOf(declaration), symbol, context)) return false;
  return rewritesOrigin(declaration, call, symbol, context);
}
