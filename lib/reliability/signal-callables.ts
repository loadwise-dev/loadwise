// Which function body an updater expression hands to a setter — an inline arrow, a named function, or a method the
// class really calls — and whether that body hands the same reference back. A member a subclass can override, or
// that the class assigns over, is not that body.
import { ts } from '../performance/engine/compiler.js';
import { isReassigned } from '../security/taint/guards.js';
import { isAsyncFunction } from '../shared/analysis/ast-helpers.js';
import { staticMemberName } from '../shared/analysis/ast-semantics.js';
import { unwrapStableAlias } from './signal-aliases.js';
import { declarationOf } from './signal-sources.js';
import { isAssignmentOperator } from './source-helpers.js';
import {
  firstSuspensionEnd,
  isAnalyzableCallable,
  isGeneratorCallable,
  isOverridableMethod,
  isSynchronousCallbackCall,
  valueParameter,
} from './signal-updater-flow.js';
import type {
  ConciseBody,
  Expression,
  MethodDeclaration,
  Node,
  PostfixUnaryExpression,
  PrefixUnaryExpression,
} from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';
import type { CallableBody } from './signal-updater-flow.js';

type SignalUpdater = CallableBody;

function isIncrementOrDecrement(node: Node): node is PrefixUnaryExpression | PostfixUnaryExpression {
  if (!ts.isPrefixUnaryExpression(node) && !ts.isPostfixUnaryExpression(node)) return false;
  return node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
}

function isSignalUpdater(node: Node): node is SignalUpdater {
  return (
    ts.isArrowFunction(node) ||
    ts.isFunctionExpression(node) ||
    ts.isFunctionDeclaration(node) ||
    ts.isMethodDeclaration(node)
  );
}

// `this.append = (previous) => [...]`, `this['append'] = …` and the same through a stable alias of `this` all
// replace the method the class declares, so the declaration no longer says what the updater returns. A subclass can
// also override any member that is not private.
function isStableMethod(declaration: MethodDeclaration, checker: CheckerAdapter): boolean {
  if (isOverridableMethod(declaration)) return false;
  const owner = declaration.parent;
  if (!ts.isClassLike(owner) || !ts.isIdentifier(declaration.name)) return false;
  const name = declaration.name.text;
  let assigned = false;
  const visit = (node: Node, directMember: boolean, reboundFunction: Node | undefined): void => {
    if (assigned) return;
    // A nested class owns its own instance, so a member write there is not a write to this class.
    if (node !== owner && ts.isClassLike(node)) return;
    // A non-arrow nested function rebinds `this`, but an alias of the class instance it closes over still writes
    // this class's member.
    const rebound =
      reboundFunction ??
      (node !== owner && !directMember && ts.isFunctionLike(node) && !ts.isArrowFunction(node) ? node : undefined);
    const target =
      ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)
        ? ts.skipOuterExpressions(node.left)
        : undefined;
    if (target && (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target))) {
      const receiver = unwrapStableAlias(target.expression, checker, target.pos);
      const reboundThis =
        rebound !== undefined &&
        receiver.kind === ts.SyntaxKind.ThisKeyword &&
        receiver.pos >= rebound.pos &&
        receiver.end <= rebound.end;
      if (staticMemberName(target) === name && receiver.kind === ts.SyntaxKind.ThisKeyword && !reboundThis) {
        assigned = true;
        return;
      }
    }
    ts.forEachChild(node, (child) => visit(child, false, rebound));
  };
  ts.forEachChild(owner, (child) => visit(child, true, undefined));
  return !assigned;
}

// An object literal the expression names still holds the method a call resolves to, as long as the binding is stable
// and no statement before the call replaces the member.
function isStableMember(owner: Expression, name: string, checker: CheckerAdapter, before: number): boolean {
  let written = false;
  const visit = (node: Node): void => {
    if (written) return;
    if (node.pos >= before) return;
    const target =
      ts.isBinaryExpression(node) && isAssignmentOperator(node.operatorToken.kind)
        ? ts.skipOuterExpressions(node.left)
        : undefined;
    if (
      target &&
      target.pos < before &&
      (ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) &&
      staticMemberName(target) === name &&
      unwrapStableAlias(target.expression, checker, target.pos) === owner
    ) {
      written = true;
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(owner.getSourceFile());
  return !written;
}

function objectLiteralMethod(
  expression: Expression,
  checker: CheckerAdapter,
  name: string,
): MethodDeclaration | undefined {
  const owner = unwrapStableAlias(expression, checker);
  if (!ts.isObjectLiteralExpression(owner)) return;
  for (const property of owner.properties) {
    if (ts.isMethodDeclaration(property) && ts.isIdentifier(property.name) && property.name.text === name) {
      if (!isStableMember(owner, name, checker, expression.pos)) return;
      return property.body ? property : undefined;
    }
  }
}

function resolveCallable(expression: Expression, checker: CheckerAdapter): CallableBody | undefined {
  const value = unwrapStableAlias(expression, checker);
  if (isSignalUpdater(value)) return value.body ? value : undefined;
  if (ts.isIdentifier(value)) {
    const symbol = checker.getSymbolAtLocation(value);
    const declaration = symbol?.valueDeclaration;
    if (
      declaration?.getSourceFile() === value.getSourceFile() &&
      symbol &&
      ts.isFunctionDeclaration(declaration) &&
      declaration.body &&
      !isReassigned(value.getSourceFile(), symbol, checker)
    ) {
      return declaration;
    }
  }
  if (ts.isPropertyAccessExpression(value) && ts.isIdentifier(value.name)) {
    if (value.expression.kind === ts.SyntaxKind.ThisKeyword) {
      const declaration = declarationOf(value.name, checker);
      if (
        declaration?.getSourceFile() === value.getSourceFile() &&
        ts.isMethodDeclaration(declaration) &&
        declaration.body &&
        isStableMethod(declaration, checker)
      )
        return declaration;
    } else {
      const method = objectLiteralMethod(value.expression, checker, value.name.text);
      if (method) return method;
    }
  }
}

function resolveUpdater(argument: Expression, checker: CheckerAdapter): SignalUpdater | undefined {
  const callable = resolveCallable(argument, checker);
  return callable && isSignalUpdater(callable) ? callable : undefined;
}

// A concise body is the parameter itself, or every `return` hands it back and the block ends with one.
function returnsParameter(body: ConciseBody, parameter: Node, checker: CheckerAdapter): boolean {
  const isParameter = (value: Expression) => {
    const name = ts.skipOuterExpressions(value);
    return ts.isIdentifier(name) && declarationOf(name, checker) === parameter;
  };
  if (!ts.isBlock(body)) return isParameter(body);
  const last = body.statements.at(-1);
  if (!last || !ts.isReturnStatement(last)) return false;
  let same = true;
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node)) {
      same &&= node.expression !== undefined && isParameter(node.expression);
    }
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return same;
}

// The function-like nodes that run while the updater runs: an immediately invoked function up to its first
// suspension, each callback a synchronous API invokes, and every callable the reached code calls by name. A closure
// nothing reaches, and a handler a scheduler holds for later, do not run during the updater.
export function synchronousCallables(body: Node, checker: CheckerAdapter): Set<Node> {
  const reached = new Set<Node>();
  const queue: Node[] = [body];
  reached.add(body);
  const enqueue = (candidate: Node | undefined): void => {
    if (!candidate || reached.has(candidate) || isGeneratorCallable(candidate)) return;
    reached.add(candidate);
    queue.push(candidate);
  };
  for (let index = 0; index < queue.length; index += 1) {
    const current = queue[index];
    const suspendAt = isAsyncFunction(current) ? firstSuspensionEnd(current) : undefined;
    const visit = (node: Node): void => {
      if ((suspendAt !== undefined && node.pos >= suspendAt) || (node !== current && ts.isFunctionLike(node))) return;
      if (ts.isCallExpression(node)) {
        enqueue(resolveCallable(node.expression, checker));
        if (isSynchronousCallbackCall(node, checker))
          for (const argument of node.arguments) enqueue(resolveCallable(argument, checker));
      }
      ts.forEachChild(node, visit);
    };
    ts.forEachChild(current, visit);
  }
  return reached;
}

function isParameterReassignedInBody(body: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  let reassigned = false;
  const reachable = synchronousCallables(body, checker);
  const walk = (node: Node, suspendAt: number | undefined): void => {
    if (reassigned || (suspendAt !== undefined && node.pos >= suspendAt)) return;
    if (node !== body && ts.isFunctionLike(node)) {
      // A nested function that runs when the updater runs can still assign the parameter it closes over; one that
      // is never called, or only runs after a suspension, cannot.
      if (!reachable.has(node)) return;
      ts.forEachChild(node, (child) => walk(child, isAsyncFunction(node) ? firstSuspensionEnd(node) : undefined));
      return;
    }
    if (ts.isIdentifier(node) && node.text === symbol.name && ts.isAssignmentTarget(node)) {
      const assigned = ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node);
      if (assigned === symbol) reassigned = true;
      return;
    }
    if (
      ts.isBinaryExpression(node) &&
      isAssignmentOperator(node.operatorToken.kind) &&
      ts.isIdentifier(ts.skipOuterExpressions(node.left)) &&
      checker.getSymbolAtLocation(ts.skipOuterExpressions(node.left)) === symbol
    ) {
      reassigned = true;
      return;
    }
    if (
      isIncrementOrDecrement(node) &&
      ts.isIdentifier(ts.skipOuterExpressions(node.operand)) &&
      checker.getSymbolAtLocation(ts.skipOuterExpressions(node.operand)) === symbol
    ) {
      reassigned = true;
    }
    ts.forEachChild(node, (child) => walk(child, suspendAt));
  };
  walk(body, undefined);
  return reassigned;
}

// The parameter an updater hands straight back, which the setter's reference comparison then sees as no change.
function sameValueUpdater(updater: SignalUpdater | undefined, checker: CheckerAdapter) {
  if (!updater?.body || !isAnalyzableCallable(updater)) return;
  const parameter = valueParameter(updater);
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return;
  const symbol = checker.getSymbolAtLocation(parameter.name);
  if (
    symbol &&
    returnsParameter(updater.body, parameter, checker) &&
    !isParameterReassignedInBody(updater.body, symbol, checker)
  )
    return parameter;
}

export { isIncrementOrDecrement, isSignalUpdater, resolveCallable, resolveUpdater, sameValueUpdater };
